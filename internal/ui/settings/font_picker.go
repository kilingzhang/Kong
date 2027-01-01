package settings

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/ui/kit"
	"kong/internal/ui/live"
	"kong/locales"
)

// fontsState is what the font pickers know of this device's fonts.
type fontsState struct {
	asked     bool
	installed []ui.FontFamily
	pick      fontPickState
}

// fontPickState is where the person is in the one picker that is open.
type fontPickState struct {
	open      string // key of the picker, "" for none
	query     string
	highlight int // a row by its place in the list, -1 for none
}

// fontPicker is a setting that picks the font of one of Kong's roles
// (kit.TextFont) from the fonts this device has.
type fontPicker struct {
	key, title, detail string
	choice             *string
	// code offers fonts for code alone.
	code bool
	// lead are the choices that are no font of the device's.
	lead     []kit.SelectOption
	onChange func()
}

// fontRow is one line of the picker: a heading, or a font to choose.
type fontRow struct {
	heading      string
	value, label string
	// suggested tells the line of a font below the first heading from the one it
	// has among all fonts.
	suggested bool
}

// starts is 1 when the font's name starts with query, which is lower case.
func (r fontRow) starts(query string) int {
	if strings.HasPrefix(strings.ToLower(r.label), query) {
		return 1
	}
	return 0
}

// suggestedFonts are those that read well as the font of the whole app, in the
// order they are offered in where they are installed.
var suggestedFonts = []string{
	"Inter", "Helvetica Neue", "Avenir Next", "Segoe UI Variable", "Segoe UI",
	"PingFang SC", "Hiragino Sans GB", "Microsoft YaHei UI", "Source Han Sans SC", "Noto Sans SC", "LXGW WenKai", "Songti SC",
}

// signFonts draw signs in place of letters.
var signFonts = []string{"Dingbats", "Webdings", "Wingdings", "Symbol", "Ornaments", "Emoji", "Braille", "MDL2", "Fluent Icons", "Bitmap"}

// installedFonts lists the fonts this device has, once the system has named
// them: the first time takes a moment, so nothing waits for it.
func (s *Controller) installedFonts() []ui.FontFamily {
	if !s.fonts.asked {
		s.fonts.asked = true
		s.listFonts(func(all []ui.FontFamily) {
			s.fonts.installed = all
			s.host.InvalidateAllWindows()
		})
	}
	return s.fonts.installed
}

// systemFonts asks the system for its fonts away from the windows.
func (s *Controller) systemFonts(done func([]ui.FontFamily)) {
	go func() {
		all := ui.FontFamilies()
		s.host.PostHubUIUpdate(func() { done(all) })
	}()
}

// offeredFonts are the fonts that suit the text of the app, or code. Fonts that
// also hold Chinese often do not say that they are for code, but their name does.
func offeredFonts(all []ui.FontFamily, code bool) []string {
	var out []string
	for _, f := range all {
		signs := slices.ContainsFunc(signFonts, func(s string) bool { return strings.Contains(f.Name, s) })
		forCode := f.Monospaced || slices.ContainsFunc(strings.Fields(f.Name), func(w string) bool { return w == "Mono" || w == "Code" })
		// The system's font for code is offered as such.
		if !signs && (!code || forCode) && f.Name != "SF Mono" {
			out = append(out, f.Name)
		}
	}
	return out
}

// fontRows are the lines of the picker for query.
func (f *fontPicker) rows(tx locales.Messages, all []ui.FontFamily, query string) []fontRow {
	query = strings.ToLower(strings.TrimSpace(query))
	var rows []fontRow
	add := func(value, label string) {
		if strings.Contains(strings.ToLower(label), query) {
			rows = append(rows, fontRow{value: value, label: label})
		}
	}
	for _, o := range f.lead {
		add(o.Value, o.Label)
	}
	names := offeredFonts(all, f.code)
	if now := strings.TrimSpace(*f.choice); now != "" && !slices.Contains(names, now) && !slices.ContainsFunc(f.lead, func(o kit.SelectOption) bool { return o.Value == f.chosen() }) {
		add(now, fontLabel(now)) // Several names, or a font this device lacks.
	}
	if !f.code && query == "" {
		var known []string
		for _, name := range suggestedFonts {
			if slices.Contains(names, name) {
				known = append(known, name)
			}
		}
		if len(known) > 0 {
			rows = append(rows, fontRow{heading: tx.FontSuggested()})
			for _, name := range known {
				rows = append(rows, fontRow{value: name, label: name, suggested: true})
			}
			rows = append(rows, fontRow{heading: tx.FontAll()})
		}
	}
	for _, name := range names {
		add(name, name)
	}
	if query != "" {
		// What starts with the words comes first.
		slices.SortStableFunc(rows, func(a, b fontRow) int { return b.starts(query) - a.starts(query) })
	}
	return rows
}

// chosen is the person's choice as the picker offers it.
func (f *fontPicker) chosen() string {
	now := strings.TrimSpace(*f.choice)
	if f.code && (now == "SF Mono" || now == kit.SystemCodeFont) {
		// What earlier versions called the system's font for code.
		if slices.ContainsFunc(f.lead, func(o kit.SelectOption) bool { return o.Value == kit.SystemCodeFont }) {
			return kit.SystemCodeFont
		}
		return ""
	}
	return now
}

// fontLabel names a choice, which can be several fonts of which the first the
// device has counts.
func fontLabel(choice string) string {
	first, _, _ := strings.Cut(choice, ",")
	return strings.TrimSpace(first)
}

// missingFont names the chosen font when the device has none of that name.
func (f *fontPicker) missing(all []ui.FontFamily) string {
	now := f.chosen()
	if len(all) == 0 || now == "" || slices.ContainsFunc(f.lead, func(o kit.SelectOption) bool { return o.Value == now }) {
		return ""
	}
	for name := range strings.SplitSeq(now, ",") {
		if slices.ContainsFunc(all, func(f ui.FontFamily) bool { return strings.EqualFold(f.Name, strings.TrimSpace(name)) }) {
			return ""
		}
	}
	return fontLabel(now)
}

// font is how name is drawn in the picker: in itself.
func (f *fontPicker) font(value string) string {
	if f.code {
		return kit.CodeFont(value)
	}
	return kit.TextFont(value)
}

func (f *fontPicker) label() string {
	now := f.chosen()
	for _, o := range f.lead {
		if o.Value == now {
			return o.Label
		}
	}
	return fontLabel(now)
}

// fontRowSetting draws the setting of f.
func (s *Controller) fontRowSetting(p kit.Palette, f fontPicker) {
	tx, st := s.host.Tx(), &s.fonts.pick
	live.Sync(func() { s.installedFonts() })
	kit.SettingsRow(p, f.title, func() string {
		if name := f.missing(s.fonts.installed); name != "" {
			return tx.FontMissingFmt(name)
		}
		return f.detail
	}, func() {
		open := live.Via(func() bool { return st.open == f.key }, func(on bool) {
			if on {
				*st = fontPickState{open: f.key, highlight: -1}
			} else if st.open == f.key {
				st.open = ""
			}
		})
		b := ui.ButtonBase().Key(f.key).Role(ui.RolePopUpButton).Label(f.title).Description(live.Of(f.label)).Expanded(open).Style(style.Width(180))
		kit.SettingsSelectLook(b, live.Of(f.label))
		b.OnClick(func() { open.Set(!open.Peek()) })
		_, _, _, _, _, _, _, popup := kit.SettingsSurfacesFor(kit.Theme())
		kit.PhonePopoverOrSheet(b, kit.PhonePopoverSheetOpts{
			Key: f.key, Open: open, Title: f.title, SheetBg: popup, BorderCol: p.Text.Alpha(.14), Place: ui.Placement{Offset: 4},
		}, func(panel ui.Element, sheet bool) {
			if !sheet {
				panel.Style(style.Width(280), style.MaxHeight(380), style.Overflow(style.Clip), style.Radius(10), style.Background(popup), style.BorderWidth(1), style.BorderColor(p.Text.Alpha(.12)),
					style.Shadow(style.BoxShadow{Y: 8, Blur: 24, Color: style.RGBA(0, 0, 0, .22)}))
			}
			fontMenu{Controller: s, fontPicker: f, p: p, tx: tx, sheet: sheet}.show()
		})
	})
}

// fontMenu is the open picker: a search, and the fonts each drawn in itself.
type fontMenu struct {
	*Controller
	fontPicker
	p     kit.Palette
	tx    locales.Messages
	sheet bool
}

func (m fontMenu) show() {
	st := &m.fonts.pick
	rows := live.Memo(func() []fontRow { return m.rows(m.tx, m.fonts.installed, st.query) })
	m.search(rows)
	live.Show(func() bool { return len(rows()) == 0 }, func() {
		ui.Text(m.tx.FontNone()).Style(style.FontSize(kit.FontBody), style.TextColor(m.p.Muted), style.Padding(10, 14, 14, 14))
	}, func() {
		// The fonts another search finds begin at the top.
		ui.DynamicOn(live.Of(func() string { return st.query }), func(query string) {
			list := live.List(rows, func(r fontRow) fontRow { return r }, func(r fontRow, at ui.ListRow) { m.line(r, at) }).
				EstimatedRowHeight(fontRowHeight(fontRow{}, m.sheet)).Role(ui.RoleListBox).Style(style.Width(style.Fill), style.Padding(5, 6), style.MinHeight(0))
			if m.sheet {
				list.Style(style.Grow(1))
			}
			if at := m.place(ui.Untrack(rows)); query == "" && at > 3 {
				list.ScrollTo(at, style.Center)
			}
			ui.Watch(live.Of(func() int { return st.highlight }), func(at, was int) {
				if at >= 0 && at != was {
					list.ScrollTo(at, 0)
				}
			})
			list.TabStop(false).FocusRing(false).ScrollbarAxes(false, !m.sheet)
		})
	})
}

// place is where the person's choice is among rows, -1 for nowhere.
func (f *fontPicker) place(rows []fontRow) int {
	return slices.IndexFunc(rows, func(r fontRow) bool { return r.heading == "" && r.value == f.chosen() })
}

func fontRowHeight(r fontRow, sheet bool) float32 {
	switch {
	case r.heading != "":
		return 26
	case sheet:
		return 46
	}
	return 28
}

func (m fontMenu) search(rows func() []fontRow) {
	st, height, size := &m.fonts.pick, float32(36), kit.FontBody
	row := ui.Row().Style(style.Width(style.Fill), style.NoShrink(true), style.Padding(0, 12), style.Gap(8))
	if m.sheet {
		height, size = 42, kit.FontHeading
		row.Style(style.Radius(10), style.Background(m.p.Text.Alpha(.06)))
	} else {
		row.Style(style.BorderColor(m.p.Text.Alpha(.10)), style.BorderWidth(0, 0, 1, 0))
	}
	row.Style(style.Height(height)).Children(func() {
		kit.SearchIcon.StandardView(m.p.Muted).Style(style.NoShrink(true))
		in := ui.TextInputBase(live.Field(func() *string { return &st.query })).Placeholder(m.tx.FontSearch()).
			OnChange(func() {
				st.highlight = -1
				if strings.TrimSpace(st.query) != "" {
					st.highlight = 0
				}
			}).
			OnTextKey(func(k ui.TextKey) bool { return m.key(rows(), k) })
		in.Label(m.tx.FontSearch()).Key("search").Style(style.Grow(1), style.MinWidth(0), style.Height(height-4), style.FontSize(size), style.TextColor(m.p.Text), style.PlaceholderColor(m.p.Tertiary))
		if !m.sheet {
			in.Focus()
		}
	})
}

// key is what the keys do in the search: the arrows move among the fonts,
// passing the headings, and Return picks.
func (m fontMenu) key(rows []fontRow, k ui.TextKey) bool {
	st, step := &m.fonts.pick, 0
	switch k.Key {
	case ui.KeyDown:
		step = 1
	case ui.KeyUp:
		step = -1
	case ui.KeyEnter:
		if st.highlight >= 0 && st.highlight < len(rows) {
			m.pick(rows[st.highlight].value)
		}
		return true
	default:
		return false
	}
	at := st.highlight
	if at < 0 {
		at = m.place(rows)
	}
	for at += step; at >= 0 && at < len(rows); at += step {
		if rows[at].heading == "" {
			st.highlight = at
			break
		}
	}
	return true
}

func (m fontMenu) pick(value string) {
	m.fonts.pick.open = ""
	if *m.choice == value {
		return
	}
	*m.choice = value
	m.onChange()
}

func (m fontMenu) line(r fontRow, at ui.ListRow) {
	height := style.Height(fontRowHeight(r, m.sheet))
	if r.heading != "" {
		ui.Row().Style(style.Width(style.Fill), height, style.Padding(0, 8, 3, 8), style.Align(style.End)).Children(func() {
			ui.Text(r.heading).Style(style.FontSize(kit.FontCaption), style.FontWeight(kit.WeightStrong), style.TextColor(m.p.Tertiary), style.SingleLine(true))
		})
		return
	}
	size, radius, lit := kit.FontBody, float32(6), style.Background(m.p.Text.Alpha(.08))
	if m.sheet {
		size, radius = kit.FontHeading, 10
	}
	chosen := live.Of(func() bool { return r.value == m.chosen() })
	row := ui.ButtonBase().Role(ui.RoleOption).Label(r.label).AccessSelected(chosen).TabStop(false).
		Style(style.Width(style.Fill), height, style.Padding(0, 10, 0, 6), style.Gap(6), style.Radius(radius), style.Justify(style.Start),
			style.When(live.Of(func() bool { return r.value == m.chosen() || m.fonts.pick.highlight == at.Index() }), lit), kit.Hovered(lit), style.Pressed(style.Background(m.p.Pressed)))
	kit.ApplyTouchPressScale(row, .985, kit.MotionContextDisabled())
	row.Children(func() {
		ui.Box().Style(style.Width(14), style.Height(14), style.NoShrink(true), style.Align(style.Center), style.Justify(style.Center)).Children(func() {
			ui.Show(chosen, func() { kit.CheckIcon.StandardView(m.p.Accent) })
		})
		own := style.Of()
		if font := m.font(r.value); font != "" {
			own = style.Font(font)
		}
		ui.Text(r.label).Style(style.FontSize(size), style.TextColor(m.p.Text), style.SingleLine(true), style.Grow(1), style.Shrink(1), style.MinWidth(0), own)
		if m.code {
			// The letters that fonts for code tell apart.
			ui.Text("0O 1lI").Style(own, style.FontSize(kit.Smaller(size)), style.TextColor(m.p.Tertiary), style.SingleLine(true), style.NoShrink(true))
		}
	})
	row.OnClick(func() { m.pick(r.value) })
}
