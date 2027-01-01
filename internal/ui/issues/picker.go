package issues

import (
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo/plugins/sfsymbols"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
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
	// at is the entry chosen now, and hover the one the pointer was on last, so
	// that a pointer at rest does not take the choice from the keys. byKeys says
	// that those made it.
	at, hover int
	byKeys    bool
	seen      string
	// sub is the entry whose own entries show, -1 for none; subAt is where the
	// keys are among them, -1 while they are not in there.
	sub, subAt int
	// came is when the pointer came to the entry it is on, until that has
	// opened its own entries or closed those of another one.
	came time.Time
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

// menuOpen reports whether a menu shows.
func (ctl *Controller) menuOpen(key string) bool {
	st := ctl.menus[key]
	return st != nil && st.open
}

// openMenu opens a menu, or closes the one that shows.
func (ctl *Controller) openMenu(key string) {
	st := ctl.menu(key)
	*st = menuState{open: !st.open, at: -1, hover: -1, sub: -1, subAt: -1, seen: "\x00"}
	if ctl.lastMenus[0] != key {
		ctl.lastMenus = [2]string{key, ctl.lastMenus[0]}
	}
}

func (ctl *Controller) closeMenu(key string) {
	if ctl.menuOpen(key) {
		ctl.menu(key).open = false
	}
}

// opens is whether a menu shows, for what draws it.
func (ctl *Controller) opens(key string) *ui.Signal[bool] {
	return live.Via(func() bool { return ctl.menuOpen(key) }, func(on bool) {
		if on {
			ctl.openMenu(key)
		} else {
			ctl.closeMenu(key)
		}
	})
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

// opener has a button open a menu, and draws that.
func (d *pen) opener(btn ui.Element, o picker) {
	btn.OnClick(func() { d.ctl.openMenu(o.key) })
	d.picker(btn, o)
}

// picker draws a menu at anchor while it is open.
func (d *pen) picker(anchor ui.Element, o picker) {
	at := ui.Placement{Offset: 6, EdgeMargin: 10}
	if o.end {
		at.Align = s.End
	}
	kit.PhonePopoverOrSheet(anchor, kit.PhonePopoverSheetOpts{
		Key: o.key, Open: d.ctl.opens(o.key), Title: o.title, SheetBg: d.surf.PopoverBg, BorderCol: d.surf.PopoverBorder, Place: at,
	}, func(panel ui.Element, sheet bool) {
		m := &picking{pen: d, picker: o, st: d.ctl.menu(o.key), sheet: sheet}
		m.items = live.Memo(func() []item { return o.items(strings.TrimSpace(m.st.find)) })
		live.Sync(m.follow)
		if sheet {
			m.showSheet()
		} else {
			m.show(panel)
		}
	})
}

// menuPanel gives a menu its look.
func (d *pen) menuPanel(panel ui.Element, w float32) ui.Element {
	return panel.Style(column, s.Width(w), s.Padding(6), s.Gap(2), s.Radius(12), s.Background(d.surf.PopoverBg), s.BorderWidth(1), s.BorderColor(d.surf.PopoverBorder),
		s.Shadow(s.BoxShadow{Y: 12, Blur: 32, Color: s.RGBA(0, 0, 0, .24)}))
}

// picking is a picker while it is open.
type picking struct {
	*pen
	picker
	st    *menuState
	items func() []item
	sheet bool
}

// entries are the entries of the one at i, none when it has none.
func (m *picking) entries(i int) []item {
	if all := m.items(); i >= 0 && i < len(all) && all[i].sub != nil {
		return all[i].sub()
	}
	return nil
}

// subGrace is how long the entries beside a menu stay while the pointer
// crosses others on its way to them.
const subGrace = 260 * time.Millisecond

// follow chooses the first entry as the text changes, so that Return takes the
// best match, and opens the entries of the one the pointer rests on.
func (m *picking) follow() {
	st, items := m.st, m.items()
	if st.seen != st.find {
		opened := st.seen == "\x00"
		st.seen, st.sub, st.at = st.find, -1, -1
		if m.field != "" && st.find != "" || opened && (m.field == "" || m.lead > 0) {
			for i, it := range items {
				if !opened && i < m.lead {
					continue
				}
				if it.pickable() && (st.at < 0 || it.check) {
					st.at = i
				}
			}
		}
	}
	if st.came.IsZero() || st.hover < 0 || st.hover >= len(items) || st.hover == st.sub {
		return
	}
	opens := items[st.hover].sub != nil
	if st.sub >= 0 {
		if left := subGrace - ui.Current().Now().Sub(st.came); left > 0 {
			live.Again(left)
			return
		}
		st.sub = -1
	}
	if opens {
		st.sub, st.subAt = st.hover, -1
	}
	st.came = time.Time{}
}

// show draws the menu in its panel.
func (m *picking) show(panel ui.Element) {
	m.menuPanel(panel, m.width)
	if m.field == "" {
		panel.Focusable().FocusRing(false).AutoFocus().OnKey(func(ev ui.KeyEvent) bool { return ev.Mods == 0 && m.key(ev.Key) })
	}
	panel.Children(func() {
		if m.field == "" {
			m.rows(0)
			return
		}
		if m.lead > 0 {
			m.rows(0, m.lead)
			m.entry(item{line: true})
		}
		m.find()
		m.rows(m.lead)
	})
}

// find is the text of a picker. It has the focus, so the keys that move among
// the entries come through it.
func (m *picking) find() {
	ui.Row().Style(wide, s.Height(30), s.Padding(0, 10), s.Gap(8), middle, stays).Children(func() {
		kit.AgentSearchIcon.DrawView(13, m.tones.Tertiary, sfsymbols.Medium, true).Style(stays)
		ui.TextInputBase(live.Field(func() *string { return &m.st.find })).Placeholder(m.field).OnTextKey(func(k ui.TextKey) bool {
			return !m.sheet && k.Mods == 0 && m.key(k.Key)
		}).Key("find").Label(m.field).AutoFocus().
			Style(s.Grow(1), s.MinWidth(0), s.FontSize(kit.FontBody), s.TextColor(m.p.Text), s.PlaceholderColor(m.tones.Tertiary))
	})
	ui.Box().Style(wide, s.Height(5), s.Padding(2, 0), stays).Children(m.rule)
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

// key does what a key does in a picker, and reports whether it does something.
func (m *picking) key(k ui.Key) bool {
	st, items := m.st, m.items()
	sub := m.entries(st.sub)
	opens := st.at >= 0 && st.at < len(items) && items[st.at].sub != nil
	switch k {
	case ui.KeyDown, ui.KeyUp:
		by := 1
		if k == ui.KeyUp {
			by = -1
		}
		st.byKeys, st.came = true, time.Time{}
		if st.subAt >= 0 {
			st.subAt = step(sub, st.subAt, by)
		} else {
			st.at, st.sub = step(items, st.at, by), -1
		}
	case ui.KeyRight:
		if !opens || st.subAt >= 0 || st.find != "" {
			return false
		}
		st.sub, st.subAt = st.at, step(m.entries(st.at), -1, 1)
	case ui.KeyLeft:
		if st.subAt < 0 {
			return false
		}
		st.sub, st.subAt, st.came = -1, -1, time.Time{}
	case ui.KeyEnter:
		find := strings.TrimSpace(st.find)
		switch {
		case st.subAt >= 0 && st.subAt < len(sub):
			m.choose(sub[st.subAt])
		case opens:
			st.sub, st.subAt = st.at, step(m.entries(st.at), -1, 1)
		case st.at >= 0 && st.at < len(items):
			m.choose(items[st.at])
		case m.enter != nil && find != "":
			st.open = false
			m.enter(find)
		}
	default:
		if m.field != "" {
			return false
		}
		i := slices.IndexFunc(items, func(it item) bool { return it.key != "" && it.pickable() && numberKeys[it.key] == k })
		if i < 0 {
			return false
		}
		m.choose(items[i])
	}
	return true
}

var numberKeys = map[string]ui.Key{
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

func (m *picking) choose(it item) {
	if !it.pickable() {
		return
	}
	if !it.keep {
		m.st.open = false
	}
	if it.do != nil {
		it.do()
	}
}

// numbered is an entry with its place among the others.
type numbered struct {
	i int
	item
}

// between are the entries from lo up to hi.
func between(items []item, lo, hi int) []numbered {
	var out []numbered
	for i := lo; i < min(hi, len(items)); i++ {
		out = append(out, numbered{i, items[i]})
	}
	return out
}

// each draws entries that follow the state, and hands every one that can be
// pressed to row.
func (d *pen) each(items func() []numbered, row func(i int, el ui.Element, it item, now func() item)) {
	live.Each(items, func(n numbered) int { return n.i }, func(i int, now func() numbered) {
		it := live.Read(now).item
		if el, ok := d.entry(it); ok {
			row(i, el, it, func() item { return now().item })
		}
	})
}

// rows draws the entries from the one at from, all of them unless it says up to
// which.
func (m *picking) rows(from int, to ...int) {
	st := m.st
	hi := 1 << 30
	if len(to) > 0 {
		hi = to[0]
	}
	ui.ScrollView().Style(wide, s.MaxHeight(pickerMaxH), s.Gap(2)).Children(func() {
		m.each(func() []numbered { return between(m.items(), from, hi) }, func(i int, row ui.Element, it item, now func() item) {
			m.hot(row, func() bool { return st.at == i || st.sub == i })
			row.OnPointerMove(func(_, _ float32) {
				if st.hover == i {
					live.Quiet()
					return
				}
				st.hover, st.at, st.subAt, st.byKeys, st.came = i, i, -1, false, ui.Current().Now()
			}).OnHover(func(in bool) {
				if !in && st.hover == i {
					st.hover = -1
				}
			})
			if it.sub == nil {
				row.OnClick(func() { m.choose(now()) })
				return
			}
			row.OnClick(func() { st.sub, st.subAt = i, -1 })
			live.Show(func() bool { return st.sub == i && st.open }, func() { m.beside(row, i, max(it.subWidth, 212)) })
		})
	})
}

// hot has a row wear the look of the chosen one, and brings it into view when
// the keys get there.
func (m *picking) hot(row ui.Element, on func() bool) {
	if m.touch {
		return
	}
	row.Style(kit.Holds(on, s.Background(m.p.Text.Alpha(.065))))
	ui.Watch(live.Of(on), func(on, _ bool) {
		if on && m.st.byKeys {
			row.ScrollIntoView(ui.ScrollIntoViewOptions{NearestContainer: true})
		}
	})
}

// beside shows the entries of an entry next to it.
func (m *picking) beside(row ui.Element, i int, w float32) {
	st := m.st
	var from ui.Element
	row.Children(func() {
		// The first entry stands as high as the one it belongs to.
		from = ui.Box().Style(s.Position(s.Absolute), s.Top(-6), s.Right(0), s.Bottom(0), s.Left(0)).PassThrough(true)
	})
	ui.AttachTo(from, ui.Placement{Side: ui.SideRight, Offset: 10, EdgeMargin: 10}, func(panel ui.Element) {
		m.menuPanel(panel, w).Children(func() {
			ui.ScrollView().Style(wide, s.MaxHeight(pickerMaxH), s.Gap(2)).Children(func() {
				m.each(func() []numbered { return between(m.entries(i), 0, 1<<30) }, func(j int, row ui.Element, _ item, now func() item) {
					m.hot(row, func() bool { return st.subAt == j })
					row.OnPointerMove(func(_, _ float32) {
						if st.subAt == j && st.hover < 0 {
							live.Quiet()
							return
						}
						st.subAt, st.hover, st.byKeys, st.came = j, -1, false, time.Time{}
					}).OnClick(func() { m.choose(now()) })
				})
			})
		})
	})
}

// entry draws one entry of a menu. A line and a heading are nothing to press.
func (d *pen) entry(it item) (row ui.Element, ok bool) {
	p := d.p
	switch {
	case it.line:
		ui.Box().Style(wide, s.Height(7), s.Padding(3, 4), stays).Children(func() {
			ui.Box().Style(wide, s.Height(.5), s.Background(p.Text.Alpha(.10)))
		})
		return ui.Element{}, false
	case it.head != "":
		ui.Row().Style(wide, s.MinHeight(24), s.Padding(4, 10), middle, stays).Children(func() {
			d.text(it.head, kit.FontCaption, kit.WeightMedium, d.tones.Tertiary).Style(gives)
		})
		return ui.Element{}, false
	}
	h, font := float32(30), kit.FontBody
	if d.touch {
		h = 44
	}
	if d.phone {
		font = kit.FontHeading
	}
	row = d.entryRow(ui.ButtonBase(), it, h, font)
	return row.TabStop(false), true
}

// entryRow makes an element an entry to press.
func (d *pen) entryRow(row ui.Element, it item, h, font float32) ui.Element {
	p := d.p
	row.Style(wide, s.Height(h), s.Padding(0, 10), s.Radius(8), s.Gap(9), s.Justify(s.Start), middle, stays,
		s.Pressed(s.Background(p.Text.Alpha(.065))), s.Disabled(s.Opacity(.25))).KeepFocus().FocusRing(false).Label(it.label).Disabled(it.off)
	if it.check || it.box != noBox {
		row.Checked(it.check || it.box == tickedBox)
	}
	return row.Children(func() {
		if it.box != noBox {
			d.checkbox(it.box == tickedBox)
		}
		if it.mark != nil {
			ui.Box().Style(square(16)).Children(it.mark)
		}
		col := p.Text
		switch {
		case it.danger:
			col = p.Danger
		case it.accent:
			col = p.Accent
		}
		d.line(it.label, font, kit.WeightRegular, col).Style(s.Grow(1), gives)
		hint := it.hint
		if hint == "" && !d.touch {
			hint = it.key
		}
		if hint != "" {
			d.line(hint, kit.FontLabel, kit.WeightRegular, d.tones.Tertiary).Style(digits, s.MaxWidth(170), stays)
		}
		if it.check {
			kit.CheckIcon.DrawView(10, p.Text, sfsymbols.Bold, false).Style(stays)
		}
		if it.sub != nil {
			forwardIcon.DrawView(9, d.tones.Tertiary, sfsymbols.Bold, true).Style(stays)
		}
	})
}

// showSheet is a menu on the phone. The entries of an entry take the place of
// the others, with a way back.
func (m *picking) showSheet() {
	st := m.st
	if m.field != "" {
		m.find()
	}
	rows := func(items func() []numbered) {
		ui.ScrollView().Style(wide, s.Grow(1), s.MinHeight(0)).Children(func() {
			ui.Column().Style(wide, s.Padding(4, 0, 12, 0), s.Gap(2)).Children(func() {
				m.each(items, func(i int, row ui.Element, _ item, now func() item) {
					row.OnClick(func() {
						if it := now(); it.sub == nil {
							m.choose(it)
						} else {
							st.sub = i
						}
					})
				})
			})
		})
	}
	back := func() { st.sub = -1 }
	kit.SwipeLevels[string]{
		At: func() string {
			if items := m.items(); st.sub >= 0 && st.sub < len(items) && items[st.sub].sub != nil {
				return items[st.sub].label
			}
			return ""
		},
		From: func(name string) (string, bool) { return "", name != "" },
		Back: back, Inset: kit.PhoneSheetPadX, Foot: live.Just(float32(0)),
		Draw: func(name string) {
			if name == "" {
				rows(func() []numbered { return between(m.items(), 0, 1<<30) })
				return
			}
			of := st.sub
			if row, ok := m.entry(item{mark: func() { backIcon.StandardView(m.tones.Secondary) }, label: name}); ok {
				row.OnClick(back)
			}
			rows(func() []numbered { return between(append([]item{{line: true}}, m.entries(of)...), 0, 1<<30) })
		},
	}.Show()
}

// hangMenu hangs a menu on an element: at a right click, or a long press on a
// touch screen.
func (d *pen) hangMenu(el ui.Element, key, title string, width float32, items func() []item) {
	if d.touch {
		el.OnLongPress(func() { d.ctl.openMenu(key) })
		d.picker(el, picker{key: key, title: title, width: width, items: func(string) []item { return items() }})
		return
	}
	d.rightMenu(el, key, width, items)
}

// rightMenu is the menu that a right click opens.
func (d *pen) rightMenu(el ui.Element, key string, width float32, items func() []item) {
	m := ui.ContextMenuBase(el, d.ctl.opens(key))
	m.Popup(func(panel ui.Element) {
		d.menuPanel(panel, width)
		d.menuItems(m, items())
	})
}

// menuItems builds entries into one of the framework's own menus.
func (d *pen) menuItems(m *ui.MenuParts, items []item) {
	for _, it := range items {
		if it.line || it.head != "" {
			d.entry(it)
			continue
		}
		it.key = ""
		if it.sub != nil {
			sub := m.Submenu()
			d.entryRow(sub.Trigger, it, 30, kit.FontBody).Style(s.Focused(s.Background(d.p.Text.Alpha(.065))))
			sub.Popup(func(panel ui.Element) {
				d.menuPanel(panel, 200)
				d.menuItems(sub, it.sub())
			})
			continue
		}
		row := d.entryRow(m.Item(), it, 30, kit.FontBody).Style(s.Focused(s.Background(d.p.Text.Alpha(.065))))
		if it.do != nil {
			row.OnClick(it.do)
		}
	}
}
