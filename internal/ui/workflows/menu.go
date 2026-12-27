package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// menuItem is a line of a menu that the page draws itself: an icon or the mark
// of a project, what it does, and at the end what it is now.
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

// sheetItems are the lines for a menu that the system or a phone draws.
func sheetItems(items []menuItem) []kit.ActionSheetItem {
	out := make([]kit.ActionSheetItem, len(items))
	for i, it := range items {
		out[i] = kit.ActionSheetItem{Label: it.label, Subtitle: it.end, Icon: it.icon, Checked: it.on, Disabled: it.off, Destructive: it.danger, Separator: it.line, Run: it.run}
	}
	return out
}

// menu opens lines under a button. On a phone they are a sheet, and in the list
// that is itself open under a button a menu of the app's.
func (d *pen) menu(c *ui.Context, btn ui.Element, key, title string, build func() []menuItem) {
	ctl := d.ctl
	if d.phone || ctl.openMenu == switchMenu {
		ctl.host.AttachMenu(c, d.p, btn, key, title, func() []kit.ActionSheetItem { return sheetItems(build()) })
		return
	}
	btn.KeepFocus().OnClick(func() {
		if ctl.openMenu == key {
			ctl.openMenu = ""
			return
		}
		ctl.openMenu, ctl.menuAt = key, -1
	})
	d.menuAt(c, btn, key, title, build)
}

// menuAt shows a menu under something while it is the open one.
func (d *pen) menuAt(c *ui.Context, anchor ui.Element, key, title string, build func() []menuItem) {
	ctl := d.ctl
	open := ctl.openMenu == key
	if !open {
		return
	}
	anchor.Background(d.p.Text.Alpha(.09))
	ui.PopoverBase(c, anchor, &open, func(panel ui.Element) {
		kit.ApplyAttachedPopoverMotion(c, panel)
		panel.Column().Margin(5, 0, 0, 0).Width(menuW).Padding(5).Radius(11).Background(d.surf.PopoverBg).Border(.5, d.p.Text.Alpha(.14)).
			Shadow(0, 8, 28, 0, ui.RGBA(15, 18, 30, .18)).Role(ui.RoleMenu).Label(title).KeepFocus()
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
			ctl.openMenu = ""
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
		c.OnWindowShortcut(0, ui.KeyEscape, func() { ctl.openMenu = "" })
		panel.Children(func() {
			ui.Scroll(c.Key("scroll")).FillWidth().MaxHeight(menuMaxH).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Children(func() {
					for i, it := range items {
						d.menuRow(c, i, it, func() { choose(it) })
					}
				})
			})
		})
	})
	if !open && ctl.openMenu == key {
		ctl.openMenu = ""
	}
}

func (d *pen) menuRow(c *ui.Context, i int, it menuItem, choose func()) {
	if it.line {
		ui.Row(c.Key(i)).FillWidth().Padding(5, 9).Shrink(0).Children(func() {
			ui.Box(c.Key("l")).Grow(1).Height(.5).Background(d.p.Text.Alpha(.14))
		})
		return
	}
	row := ui.ButtonBase(c.Key(i)).FillWidth().Height(kit.TouchReach(c, 28)).Padding(0, 9).Radius(6).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		Role(ui.RoleMenuItem).KeepFocus().FocusRing(false).Label(it.label).AccessSelected(it.on).Disabled(it.off)
	if kit.TouchHover(c, row) {
		d.ctl.menuAt = i
	}
	if d.ctl.menuAt == i && !it.off || row.Pressed() {
		row.Background(d.p.Text.Alpha(.07))
	}
	if it.off {
		row.Opacity(.5)
	}
	tone := d.p.Text
	if it.danger {
		tone = d.p.Danger
	}
	row.OnClick(choose).Children(func() {
		switch {
		case it.mono != "":
			d.monogram(c, it.mono, 15)
		case it.icon != nil:
			ui.Box(c.Key("i")).Size(15, 15).Center().Shrink(0).Children(func() { it.icon.DrawView(c, 13, tone, sfsymbols.Medium, true) })
		}
		d.line(c, it.label, kit.FontBody, kit.WeightRegular, tone).Grow(1).Basis(0).MinWidth(0)
		if it.end != "" {
			d.line(c, it.end, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0).MaxWidth(110)
		}
		if it.on {
			doneIcon.DrawView(c, 12, d.p.Accent, sfsymbols.Bold, true).Shrink(0)
		}
	})
}
