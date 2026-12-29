package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// The menus of the page look alike, whether a button opens them or the other
// button of the mouse on a row. On a phone they are sheets from below.

// menuItem is a line of a menu: an icon or the mark of a project, what it does,
// and at the end what it is now.
type menuItem struct {
	icon   *kit.IconRef
	mono   string
	label  string
	end    string
	on     bool
	off    bool
	danger bool
	line   bool
	run    func()
}

const (
	menuW    = float32(236)
	menuMaxH = float32(440)
)

// sheetItems are the lines for the sheet of a phone.
func sheetItems(items []menuItem) []kit.ActionSheetItem {
	out := make([]kit.ActionSheetItem, len(items))
	for i, it := range items {
		out[i] = kit.ActionSheetItem{Label: it.label, Subtitle: it.end, Icon: it.icon, Checked: it.on, Disabled: it.off, Destructive: it.danger, Separator: it.line, Run: it.run}
	}
	return out
}

// slot says which menu is open: in the list that is itself open under a button,
// one more on top of it.
func (d *pen) slot() *string {
	if d.nested {
		return &d.ctl.innerMenu
	}
	return &d.ctl.openMenu
}

// menu opens lines under a button.
func (d *pen) menu(c *ui.Context, btn ui.Element, key, title string, build func() []menuItem) {
	ctl, slot := d.ctl, d.slot()
	if d.phone || kit.IsPhoneWorkspace(c) {
		ctl.host.AttachMenu(c, d.p, btn, key, title, func() []kit.ActionSheetItem { return sheetItems(build()) })
		return
	}
	btn.KeepFocus().OnClick(func() {
		if *slot == key {
			*slot = ""
			return
		}
		*slot, ctl.menuAt = key, -1
	})
	d.menuAt(c, btn, key, title, build)
}

// rowMenu opens lines at the pointer when a row is pressed with the other button
// of the mouse, or below the row from the keyboard.
func (d *pen) rowMenu(c *ui.Context, row ui.Element, key, title string, build func() []menuItem) {
	ctl := d.ctl
	if d.phone || kit.IsPhoneWorkspace(c) {
		ctl.host.AttachContextMenu(c, d.p, row, key, title, func() []kit.ActionSheetItem { return sheetItems(build()) })
		return
	}
	was := ctl.rightMenu == key
	open := was
	m := ui.ContextMenuBase(c, row, &open)
	var items []menuItem
	if open {
		items = build()
		open = len(items) > 0
	}
	m.Popup(func(panel ui.Element) {
		d.menuPanel(c, panel, title).MaxHeight(menuMaxH)
		for i, it := range items {
			if it.line {
				d.menuLine(c, i)
				continue
			}
			line := m.Item().Key(i).Disabled(it.off)
			d.menuRow(c, line, it, line.Highlighted())
			if line.Clicked() && it.run != nil {
				it.run()
			}
		}
	})
	switch {
	case open:
		ctl.rightMenu = key
	case was:
		ctl.rightMenu = ""
	}
}

// menuPanel gives a menu its look.
func (d *pen) menuPanel(c *ui.Context, panel ui.Element, title string) ui.Element {
	kit.ApplyAttachedPopoverMotion(c, panel)
	return panel.Column().Width(menuW).Padding(5).Radius(11).Background(d.surf.PopoverBg).Border(.5, d.p.Text.Alpha(.14)).
		Shadow(0, 8, 28, 0, ui.RGBA(15, 18, 30, .18)).Role(ui.RoleMenu).Label(title)
}

// menuAt shows a menu under something while it is the open one.
func (d *pen) menuAt(c *ui.Context, anchor ui.Element, key, title string, build func() []menuItem) {
	ctl, slot := d.ctl, d.slot()
	open := *slot == key
	if !open {
		return
	}
	anchor.Background(d.p.Text.Alpha(.09))
	ui.PopoverBase(c, anchor, &open, func(panel ui.Element) {
		d.menuPanel(c, panel, title).Margin(5, 0, 0, 0).KeepFocus()
		items := build()
		step := func(by int) {
			for range items {
				ctl.menuAt = (ctl.menuAt + by + len(items)) % len(items)
				if it := items[ctl.menuAt]; !it.line && !it.off {
					return
				}
			}
		}
		choose := func(it menuItem) {
			*slot = ""
			if it.run != nil {
				it.run()
			}
		}
		c.OnWindowShortcut(0, ui.KeyDown, func() { step(1) })
		c.OnWindowShortcut(0, ui.KeyUp, func() { step(-1) })
		c.OnWindowShortcut(0, ui.KeyEnter, func() {
			if at := ctl.menuAt; at >= 0 && at < len(items) && !items[at].off {
				choose(items[at])
			}
		})
		c.OnWindowShortcut(0, ui.KeyEscape, func() { *slot = "" })
		panel.Children(func() {
			ui.Scroll(c.Key("scroll")).FillWidth().MaxHeight(menuMaxH).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Children(func() {
					for i, it := range items {
						if it.line {
							d.menuLine(c, i)
							continue
						}
						row := ui.ButtonBase(c.Key(i)).Role(ui.RoleMenuItem).KeepFocus().FocusRing(false).Disabled(it.off)
						if kit.TouchHover(c, row) {
							ctl.menuAt = i
						}
						d.menuRow(c, row, it, ctl.menuAt == i || row.Pressed()).OnClick(func() { choose(it) })
					}
				})
			})
		})
	})
	if !open && *slot == key {
		*slot = ""
	}
}

// menuLine parts the lines of a menu.
func (d *pen) menuLine(c *ui.Context, i int) {
	ui.Row(c.Key(i)).FillWidth().Padding(5, 9).Shrink(0).Children(func() {
		ui.Box(c.Key("l")).Grow(1).Height(.5).Background(d.p.Text.Alpha(.14))
	})
}

// menuRow is a line of a menu. lit says that the pointer or the keys are on it.
func (d *pen) menuRow(c *ui.Context, row ui.Element, it menuItem, lit bool) ui.Element {
	row.FillWidth().Height(kit.TouchReach(c, 28)).Padding(0, 9).Radius(6).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		Label(it.label).Checked(it.on)
	if lit && !it.off {
		row.Background(d.p.Text.Alpha(.07))
	}
	if it.off {
		row.Opacity(.5)
	}
	tone := d.p.Text
	if it.danger {
		tone = d.p.Danger
	}
	return row.Children(func() {
		switch {
		case it.mono != "":
			d.monogram(c, it.mono, 15)
		case it.icon != nil:
			ui.Box(c.Key("i")).Size(15, 15).Center().Shrink(0).Children(func() { it.icon.DrawView(c, 13, tone, sfsymbols.Medium, true) })
		}
		d.line(c, it.label, kit.FontBody, kit.WeightRegular, tone).Grow(1).Basis(0).MinWidth(0)
		if it.end != "" {
			row.DescribedBy(d.line(c, it.end, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0).MaxWidth(110))
		}
		if it.on {
			doneIcon.DrawView(c, 12, d.p.Accent, sfsymbols.Bold, true).Shrink(0)
		}
	})
}
