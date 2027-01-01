package workflows

import (
	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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

// opens is whether the menu of a key is the open one of a slot.
func opens(slot *string, key string) *ui.Signal[bool] {
	return live.Via(func() bool { return *slot == key }, func(on bool) {
		if on {
			*slot = key
		} else if *slot == key {
			*slot = ""
		}
	})
}

// menu opens lines under a button.
func (d *pen) menu(btn ui.Element, key, title string, build func() []menuItem) {
	if d.phone || kit.IsPhoneWorkspace() {
		d.ctl.host.AttachMenu(d.p, btn, key, title, func() []kit.ActionSheetItem { return sheetItems(build()) })
		return
	}
	open := opens(d.slot(), key)
	btn.KeepFocus().Style(s.When(open.Get, s.Background(d.p.Text.Alpha(.09))))
	d.menuLines(btn.MenuBase(open), title, build, ui.Placement{Offset: 5})
}

// rowMenu opens lines at the pointer when a row is pressed with the other button
// of the mouse, or below the row from the keyboard.
func (d *pen) rowMenu(row ui.Element, key, title string, build func() []menuItem) {
	ctl := d.ctl
	if d.phone || kit.IsPhoneWorkspace() {
		ctl.host.AttachContextMenu(d.p, row, key, title, func() []kit.ActionSheetItem { return sheetItems(build()) })
		return
	}
	open := live.Via(func() bool { return ctl.rightMenu == key }, func(on bool) {
		switch {
		case !on && ctl.rightMenu == key:
			ctl.rightMenu = ""
		case on && len(build()) > 0:
			ctl.rightMenu = key
		}
	})
	d.menuLines(ui.ContextMenuBase(row, open), title, build)
}

// menuLines gives a menu its look and its lines.
func (d *pen) menuLines(m *ui.MenuParts, title string, build func() []menuItem, at ...ui.Placement) {
	m.Popup(func(panel ui.Element) {
		kit.ApplyAttachedPopoverMotion(panel)
		panel.Label(title).Style(s.Direction(s.Vertical), s.Width(menuW), s.Radius(11), s.Overflow(s.Clip), s.Background(d.surf.PopoverBg),
			s.BorderWidth(.5), s.BorderColor(d.p.Text.Alpha(.14)), s.Shadow(s.BoxShadow{Y: 8, Blur: 28, Color: s.RGBA(15, 18, 30, .18)}))
		ui.ScrollView().Style(wide, s.MaxHeight(menuMaxH)).Children(func() {
			ui.Column().Style(wide, s.Padding(5)).Children(func() {
				for _, it := range build() {
					if it.line {
						ui.Box().Style(wide, s.Padding(5, 9), stays).Children(func() {
							ui.Box().Style(wide, s.Height(.5), s.Background(d.p.Text.Alpha(.14)))
						})
						continue
					}
					d.menuRow(m.Item(), it)
				}
			})
		})
	}, at...)
}

// menuRow is a line of a menu. The one the pointer or the keys are on has the
// focus.
func (d *pen) menuRow(row ui.Element, it menuItem) {
	tone := d.p.Text
	if it.danger {
		tone = d.p.Danger
	}
	row.Style(wide, s.Height(kit.TouchReach(28)), s.Padding(0, 9), s.Radius(6), s.Gap(9), middle, stays, s.Focused(s.Background(d.p.Text.Alpha(.07))), s.Disabled(s.Opacity(.25))).
		FocusRing(false).Label(it.label).Checked(it.on).Disabled(it.off)
	if it.run != nil {
		row.OnClick(it.run)
	}
	row.Children(func() {
		switch {
		case it.mono != "":
			d.monogram(it.mono, 15)
		case it.icon != nil:
			d.mark(15, 15, *it.icon, 13, tone)
		}
		d.line(it.label, kit.FontBody, kit.WeightRegular, tone).Style(takesRest)
		if it.end != "" {
			row.DescribedBy(d.line(it.end, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(stays, s.MaxWidth(110)))
		}
		if it.on {
			doneIcon.DrawView(12, d.p.Accent, sfsymbols.Bold, true).Style(stays)
		}
	})
}
