package issues

import (
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
)

// item is one entry of a menu or a picker.
type item struct {
	// mark draws what stands before the label, in a box of 16.
	mark  func()
	label string
	hint  string
	// check marks the value that is set; box is a check box, ticked or not.
	check bool
	box   box
	// danger is for what takes something away, accent for what stands out, and
	// off for what cannot be chosen now.
	danger, accent, off bool
	// sub are the entries that open beside this one, subWidth wide where the
	// usual width is not enough.
	sub      func() []item
	subWidth float32
	do       func()
	// keep leaves the menu open once the entry is chosen.
	keep bool
	// key is the number that chooses the entry, with 0 as "0" and none as "".
	key string
	// line is a line across in place of an entry, and head a quiet heading.
	line bool
	head string
}

type box int

const (
	noBox box = iota
	emptyBox
	tickedBox
)

func ticked(on bool) box {
	if on {
		return tickedBox
	}
	return emptyBox
}

func (it item) pickable() bool { return !it.line && it.head == "" && !it.off }

// menuState is what a menu keeps while it is open.
type menuState struct {
	open bool
	find string
	// at is the entry the keys are on, and hover the one the pointer was on
	// last, so that a pointer at rest does not take the choice from the keys.
	at, hover int
	seen      string
	// sub is the entry whose own entries show, -1 for none; subAt is where the
	// keys are among them, -1 while they are not in there.
	sub, subAt int
	leaving    time.Time
	// swipe is how far a finger has pulled those entries aside on the phone.
	swipe ui.Point
}

func (ctl *Controller) menu(key string) *menuState {
	st := ctl.menus[key]
	if st == nil {
		if len(ctl.menus) > 64 {
			for k, o := range ctl.menus {
				if !o.open {
					delete(ctl.menus, k)
				}
			}
		}
		st = &menuState{}
		ctl.menus[key] = st
	}
	return st
}

// openMenu opens a menu, or closes the one that shows.
func (ctl *Controller) openMenu(key string) {
	st := ctl.menu(key)
	*st = menuState{open: !st.open, at: -1, hover: -1, sub: -1, subAt: -1, seen: "\x00"}
}

// anyMenu reports whether a menu is open, which then has the keys.
func (ctl *Controller) anyMenu() bool {
	for _, st := range ctl.menus {
		if st.open {
			return true
		}
	}
	return false
}

// picker is a menu at an element: a popover on a computer, a sheet on a phone.
type picker struct {
	key string
	// title heads the sheet.
	title string
	width float32
	// field is the hint of a field to type in, "" for none, and enter what
	// Return does with the text when no entry is chosen.
	field string
	enter func(find string)
	// items are the entries for what was typed. The first lead of them stand
	// above the field, whatever is typed.
	items func(find string) []item
	lead  int
	// end lines the menu up with the end of the element.
	end bool
}

const pickerMaxH = 380

// picker draws a menu at anchor while it is open.
func (d *pen) picker(c *ui.Context, anchor ui.Element, o picker) {
	st := d.ctl.menu(o.key)
	if !st.open && !kit.PhoneSheetShown(c, o.key) {
		return
	}
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{
		Key: o.key, Open: &st.open, Title: o.title, SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder,
	}, func(panel ui.Element, sheet bool) {
		if sheet {
			d.pickerSheet(c, o, st)
			return
		}
		items := d.pickerItems(o, st)
		if o.end {
			panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd)
		}
		panel.Margin(6, 0, 0, 0).AttachEdgeMargin(10).Label(o.title)
		d.menuPanel(panel, o.width)
		keys := d.pickerKeys(c, o, st, items)
		if o.field == "" {
			panel.Focusable().FocusRing(false).AutoFocus()
			for key, do := range keys {
				panel.OnShortcut(0, key, do)
			}
		}
		panel.Children(func() {
			if o.field != "" {
				if o.lead > 0 {
					d.pickerRows(c, "lead", st, items, 0, o.lead)
					d.entry(c, "lead-line", item{line: true}, false)
				}
				d.pickerField(c, o, st, keys)
			}
			d.pickerRows(c, "rows", st, items, o.lead, len(items))
		})
	})
}

// menuPanel gives a menu its look.
func (d *pen) menuPanel(panel ui.Element, w float32) ui.Element {
	return panel.Width(w).Padding(6).Gap(2).Radius(12).Background(d.surf.PopoverBg).Border(1, d.surf.PopoverBorder).
		Shadow(0, 12, 32, 0, ui.RGBA(0, 0, 0, .24))
}

// pickerItems lists the entries. The first one is chosen as the text changes,
// so that Return takes the best match.
func (d *pen) pickerItems(o picker, st *menuState) []item {
	items := o.items(strings.TrimSpace(st.find))
	if st.seen != st.find {
		opened := st.seen == "\x00"
		st.seen, st.sub, st.at = st.find, -1, -1
		if o.field != "" && st.find != "" || opened && (o.field == "" || o.lead > 0) {
			for i, it := range items {
				if !opened && i < o.lead {
					continue
				}
				if it.pickable() && (st.at < 0 || it.check) {
					st.at = i
				}
			}
		}
	}
	return items
}

// pickerField is the text of a picker. It has the focus, so the keys that move
// among the entries come through it.
func (d *pen) pickerField(c *ui.Context, o picker, st *menuState, keys map[ui.Key]func()) {
	p := d.p
	ui.Row(c.Key("field")).FillWidth().Height(30).Padding(0, 10).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
		kit.AgentSearchIcon.DrawView(c, 13, d.tones.Tertiary, sfsymbols.Medium, true).Shrink(0)
		ui.TextInputBase(c.Key("find"), &st.find).Grow(1).MinWidth(0).FontSize(kit.FontBody).TextColor(p.Text).
			Placeholder(o.field).PlaceholderColor(d.tones.Tertiary).Label(o.field).AutoFocus().
			OnTextKey(func(k ui.TextKey) bool {
				do := keys[k.Key]
				if do == nil || k.Mods != 0 {
					return false
				}
				do()
				return true
			})
	})
	ui.Box(c.Key("field-line")).FillWidth().Height(5).Padding(2, 0).Shrink(0).Children(func() { d.rule(c, "line") })
}

// step moves the choice up or down among entries that can be chosen, round
// from the last to the first.
func step(items []item, at, by int) int {
	n := len(items)
	for i := 1; i <= n; i++ {
		next := at + by*i
		if at < 0 && by < 0 {
			next = n - i
		}
		if next = (next%n + n) % n; items[next].pickable() {
			return next
		}
	}
	return at
}

// pickerKeys are what the keys do in a picker.
func (d *pen) pickerKeys(c *ui.Context, o picker, st *menuState, items []item) map[ui.Key]func() {
	subItems := func() []item {
		if st.sub >= 0 && st.sub < len(items) && items[st.sub].sub != nil {
			return items[st.sub].sub()
		}
		return nil
	}
	move := func(by int) {
		if st.subAt >= 0 {
			st.subAt = step(subItems(), st.subAt, by)
			return
		}
		st.at, st.sub = step(items, st.at, by), -1
	}
	enter := func() {
		if sub := subItems(); st.subAt >= 0 && st.subAt < len(sub) {
			d.choose(c, st, sub[st.subAt])
			return
		}
		if st.at < 0 || st.at >= len(items) {
			if o.enter != nil && strings.TrimSpace(st.find) != "" {
				st.open = false
				o.enter(strings.TrimSpace(st.find))
			}
			return
		}
		if items[st.at].sub != nil {
			st.sub, st.subAt = st.at, step(items[st.at].sub(), -1, 1)
			return
		}
		d.choose(c, st, items[st.at])
	}
	keys := map[ui.Key]func(){ui.KeyDown: func() { move(1) }, ui.KeyUp: func() { move(-1) }, ui.KeyEnter: enter}
	if st.at >= 0 && st.at < len(items) && items[st.at].sub != nil && st.subAt < 0 && st.find == "" {
		keys[ui.KeyRight] = enter
	}
	if st.subAt >= 0 {
		keys[ui.KeyLeft] = func() { st.sub, st.subAt = -1, -1 }
	}
	if o.field == "" {
		for _, it := range items {
			if it.key != "" && it.pickable() {
				keys[digits[it.key]] = func() { d.choose(c, st, it) }
			}
		}
	}
	return keys
}

var digits = map[string]ui.Key{
	"0": ui.Key0, "1": ui.Key1, "2": ui.Key2, "3": ui.Key3, "4": ui.Key4,
	"5": ui.Key5, "6": ui.Key6, "7": ui.Key7, "8": ui.Key8, "9": ui.Key9,
}

// digit is the number that chooses the entry at i, "" past the ninth.
func digit(i int) string {
	if i < 0 || i > 9 {
		return ""
	}
	return itoa(int64(i))
}

func (d *pen) choose(c *ui.Context, st *menuState, it item) {
	if !it.pickable() {
		return
	}
	if !it.keep {
		st.open = false
	}
	if it.do != nil {
		it.do()
	}
	c.Invalidate()
}

// subGrace is how long the entries beside a menu stay while the pointer
// crosses others on its way to them.
const subGrace = 260 * time.Millisecond

// pickerRows draws the entries from lo up to hi.
func (d *pen) pickerRows(c *ui.Context, key string, st *menuState, items []item, lo, hi int) {
	ui.Scroll(c.Key(key)).FillWidth().MaxHeight(pickerMaxH).Gap(2).Children(func() {
		for i := lo; i < hi; i++ {
			it := items[i]
			row := d.entry(c, i, it, i == st.at || i == st.sub)
			if row == (ui.Element{}) {
				continue
			}
			if row.Hovered() {
				if st.hover != i {
					st.hover, st.at, st.subAt, st.leaving = i, i, -1, c.Now()
				}
				switch {
				case it.sub != nil && st.sub != i && (st.sub < 0 || c.Now().Sub(st.leaving) >= subGrace):
					st.sub, st.subAt = i, -1
				case st.sub >= 0 && st.sub != i:
					if left := subGrace - c.Now().Sub(st.leaving); left > 0 {
						c.After(left)
					} else {
						st.sub = -1
					}
				}
			} else if st.hover == i {
				st.hover = -1
			}
			if it.sub != nil {
				row.OnClick(func() { st.sub, st.subAt = i, -1 })
				d.pickerSub(c, row, st, i, it)
				continue
			}
			row.OnClick(func() { d.choose(c, st, it) })
		}
	})
}

// pickerSub shows the entries of an entry beside it.
func (d *pen) pickerSub(c *ui.Context, row ui.Element, st *menuState, i int, it item) {
	open := st.sub == i && st.open
	if !open {
		return
	}
	ui.PopoverBase(c, row, &open, func(panel ui.Element) {
		panel.AttachTo(row, ui.AnchorTopEnd, ui.AnchorTopStart).Margin(-6, 0, 0, 10).AttachEdgeMargin(10).KeepFocus()
		d.menuPanel(panel, max(it.subWidth, 212))
		panel.Children(func() {
			ui.Scroll(c.Key("rows")).FillWidth().MaxHeight(pickerMaxH).Gap(2).Children(func() {
				for j, s := range it.sub() {
					e := d.entry(c, j, s, j == st.subAt)
					if e == (ui.Element{}) {
						continue
					}
					if e.Hovered() {
						st.subAt, st.hover, st.leaving = j, -1, c.Now()
					}
					e.OnClick(func() { d.choose(c, st, s) })
				}
			})
		})
	})
}

// entry draws one entry of a menu. It returns no element for a line or a
// heading.
func (d *pen) entry(c *ui.Context, key any, it item, hot bool) ui.Element {
	p := d.p
	switch {
	case it.line:
		ui.Box(c.Key(key)).FillWidth().Height(7).Padding(3, 4).Shrink(0).Children(func() {
			ui.Box(c.Key("line")).FillWidth().Height(0.5).Background(p.Text.Alpha(.10))
		})
		return ui.Element{}
	case it.head != "":
		ui.Row(c.Key(key)).FillWidth().MinHeight(24).Padding(4, 10).AlignItems(ui.Center).Shrink(0).Children(func() {
			d.text(c, it.head, kit.FontCaption, kit.WeightMedium, d.tones.Tertiary).MinWidth(0).Shrink(1)
		})
		return ui.Element{}
	}
	h, font := float32(30), kit.FontBody
	if d.touch {
		h = 44
	}
	if d.phone {
		font = kit.FontHeading
	}
	row := ui.ButtonBase(c.Key(key)).FillWidth().Height(h).Padding(0, 10).Radius(8).Gap(9).Justify(ui.Start).AlignItems(ui.Center).Shrink(0).
		KeepFocus().TabStop(false).FocusRing(false).Label(it.label)
	switch {
	case it.off:
		row.Disabled(true).Opacity(.5)
	case hot && !d.touch || row.Pressed():
		row.Background(p.Text.Alpha(.065))
	}
	return row.Children(func() {
		if it.box != noBox {
			d.checkbox(c, "box", it.box == tickedBox)
		}
		if it.mark != nil {
			ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(it.mark)
		}
		col := p.Text
		switch {
		case it.danger:
			col = p.Danger
		case it.accent:
			col = p.Accent
		}
		d.line(c, it.label, font, kit.WeightRegular, col).Grow(1).Shrink(1).MinWidth(0)
		hint := it.hint
		if hint == "" && !d.touch {
			hint = it.key
		}
		if hint != "" {
			d.line(c, hint, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).FontFeatures("tnum").MaxWidth(170).Shrink(0)
		}
		if it.check {
			kit.CheckIcon.DrawView(c, 10, p.Text, sfsymbols.Bold, false).Shrink(0)
		}
		if it.sub != nil {
			forwardIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Bold, true).Shrink(0)
		}
	})
}

// pickerSheet is a menu on the phone. The entries of an entry take the place of
// the others, with a way back.
func (d *pen) pickerSheet(c *ui.Context, o picker, st *menuState) {
	items := d.pickerItems(o, st)
	if o.field != "" {
		d.pickerField(c, o, st, nil)
	}
	st.at = -1
	back := func() { st.sub = -1 }
	part := func(show []item) func() {
		return func() {
			ui.Scroll(c.Key("rows")).FillWidth().Grow(1).MinHeight(0).Children(func() {
				ui.Column(c.Key("col")).FillWidth().Padding(4, 0, 12, 0).Gap(2).Children(func() {
					for i, it := range show {
						row := d.entry(c, i, it, false)
						if row == (ui.Element{}) {
							continue
						}
						row.OnClick(func() {
							if it.sub != nil {
								st.sub = i
								return
							}
							d.choose(c, st, it)
						})
					}
				})
			})
		}
	}
	level, draw := kit.SwipeLevel{Key: "part", Inset: kit.PhoneSheetPadX}, part(items)
	if st.sub >= 0 && st.sub < len(items) && items[st.sub].sub != nil {
		of := items[st.sub]
		level.Name, level.Back, level.Under = "sub", back, draw
		draw = func() {
			d.entry(c, "back", item{mark: func() { backIcon.StandardView(c, d.tones.Secondary) }, label: of.label}, false).OnClick(back)
			part(append([]item{{line: true}}, of.sub()...))()
		}
	}
	kit.BackSwipe{Offset: &st.swipe}.Level(c, level, draw)
}

// menuItems builds entries into one of the framework's own menus, as a right
// click opens it.
func (d *pen) menuItems(c *ui.Context, m ui.MenuParts, items []item) {
	p := d.p
	for i, it := range items {
		if it.line || it.head != "" {
			d.entry(c, i, it, false)
			continue
		}
		make := m.Item
		switch {
		case it.sub != nil:
			make = m.SubmenuItem
		case it.check:
			make = func() ui.Element { return m.RadioItem(true) }
		}
		row := make().FillWidth().Height(30).Padding(0, 10).Radius(8).Gap(9).AlignItems(ui.Center).Shrink(0).Label(it.label)
		if it.off {
			row.Disabled(true).Opacity(.5)
		} else if row.Highlighted() {
			row.Background(p.Text.Alpha(.065))
		}
		row.Children(func() {
			if it.mark != nil {
				ui.Box(c.Key("mark")).Size(16, 16).Center().Shrink(0).Children(it.mark)
			}
			col := p.Text
			if it.danger {
				col = p.Danger
			}
			d.line(c, it.label, kit.FontBody, kit.WeightRegular, col).Grow(1).Shrink(1).MinWidth(0)
			if it.hint != "" {
				d.line(c, it.hint, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Shrink(0)
			}
			if it.check {
				kit.CheckIcon.DrawView(c, 10, p.Text, sfsymbols.Bold, false).Shrink(0)
			}
			if it.sub != nil {
				forwardIcon.DrawView(c, 9, d.tones.Tertiary, sfsymbols.Bold, true).Shrink(0)
			}
		})
		if it.sub != nil {
			m.Submenu(row, func(panel ui.Element) {
				d.menuPanel(panel, 200)
				d.menuItems(c, m, it.sub())
			})
			continue
		}
		if row.Clicked() && it.do != nil {
			it.do()
		}
	}
}
