package settings

import (
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
	"kong/internal/ui/kit"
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
	focus     bool
	list      ui.ListState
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
				add(name, name)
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
func (s *Controller) fontRowSetting(c *ui.Context, p kit.Palette, f fontPicker) {
	tx, all := s.host.Tx(c), s.installedFonts()
	detail := f.detail
	if name := f.missing(all); name != "" {
		detail = tx.FontMissingFmt(name)
	}
	kit.SettingsRow(c, p, f.title, detail, func() {
		st := &s.fonts.pick
		open := st.open == f.key
		b := ui.ButtonBase(c.Key(f.key)).Role(ui.RolePopUpButton).Label(f.title).Description(f.label()).Expanded(open).Width(180)
		kit.SettingsSelectLook(c, b, f.label())
		b.OnClick(func() {
			if st.open == f.key {
				st.open = ""
				return
			}
			*st = fontPickState{open: f.key, highlight: -1, focus: true}
			rows := f.rows(tx, all, "")
			if at := slices.IndexFunc(rows, func(r fontRow) bool { return r.heading == "" && r.value == f.chosen() }); at > 3 {
				st.list.ScrollTo(at, ui.Center)
			}
		})
		if open || kit.PhoneSheetShown(c, f.key) {
			s.fontMenu(c, p, f, b, all)
		}
	})
}

// fontMenu is the open picker: a search, and the fonts each drawn in itself.
func (s *Controller) fontMenu(c *ui.Context, p kit.Palette, f fontPicker, anchor ui.Element, all []ui.FontFamily) {
	t, tx, st := c.Theme(), s.host.Tx(c), &s.fonts.pick
	_, _, _, _, _, _, _, popup := kit.SettingsSurfacesFor(t)
	open := st.open == f.key
	kit.PhonePopoverOrSheet(c, anchor, kit.PhonePopoverSheetOpts{Key: f.key, Open: &open, Title: f.title, SheetBg: popup, BorderCol: t.Text.Alpha(.14)}, func(panel ui.Element, sheet bool) {
		c.OnWindowShortcut(0, ui.KeyEscape, func() { st.open = "" })
		rows := f.rows(tx, all, st.query)
		if !sheet {
			panel.Column().Clip().Margin(4, 0, 0, 0).Width(280).MaxHeight(380).Radius(10).Background(popup).Border(1, t.Text.Alpha(.12)).
				Shadow(0, 8, 24, 0, ui.RGBA(0, 0, 0, .22)).Label(f.title)
		}
		s.fontSearch(c, p, f, rows, sheet)
		if len(rows) == 0 {
			ui.Text(c, tx.FontNone()).FontSize(kit.FontBody).TextColor(p.Muted).Padding(10, 14, 14, 14)
			return
		}
		height := float32(10)
		for _, r := range rows {
			height += fontRowHeight(r, sheet)
		}
		list := ui.List(c.Key(f.key+"-list"), &st.list, len(rows), func(i int) { s.fontLine(c, p, f, rows[i], i, sheet) }).
			FillWidth().Padding(5, 6).MinHeight(0).Shrink(1).Role(ui.RoleListBox).ScrollbarAxes(false, !sheet)
		if sheet {
			list.Grow(1)
		} else {
			list.Height(height)
		}
	})
	if !open && st.open == f.key {
		st.open = ""
	}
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

func (s *Controller) fontSearch(c *ui.Context, p kit.Palette, f fontPicker, rows []fontRow, sheet bool) {
	tx, st, t := s.host.Tx(c), &s.fonts.pick, c.Theme()
	height, size := float32(36), kit.FontBody
	row := ui.Row(c.Key(f.key+"-search-box")).FillWidth().Shrink(0).Padding(0, 12).Gap(8).AlignItems(ui.Center)
	if sheet {
		height, size = 42, kit.FontHeading
		row.Radius(10).Background(t.Text.Alpha(.06))
	} else {
		row.BorderWidth(0, 0, 1, 0).BorderColor(t.Text.Alpha(.10))
	}
	row.Height(height).Children(func() {
		kit.SearchIcon.StandardView(c, p.Muted).Shrink(0)
		in := ui.TextInputBase(c.Key(f.key+"-search"), &st.query).Grow(1).MinWidth(0).Height(height - 4).FontSize(size).
			TextColor(p.Text).PlaceholderColor(p.Tertiary).Placeholder(tx.FontSearch()).Label(tx.FontSearch())
		if st.focus && !sheet {
			st.focus = false
			in.Focus()
		}
		in.OnChange(func() {
			st.highlight, st.list = -1, ui.ListState{}
			if strings.TrimSpace(st.query) != "" {
				st.highlight = 0
			}
		})
		in.OnTextKey(func(k ui.TextKey) bool { return s.fontKey(f, rows, k) })
	})
}

// fontKey is what the keys do in the search: the arrows move among the fonts,
// passing the headings, and Return picks.
func (s *Controller) fontKey(f fontPicker, rows []fontRow, k ui.TextKey) bool {
	st, step := &s.fonts.pick, 0
	switch k.Key {
	case ui.KeyDown:
		step = 1
	case ui.KeyUp:
		step = -1
	case ui.KeyEnter:
		if st.highlight >= 0 && st.highlight < len(rows) {
			s.pickFont(f, rows[st.highlight].value)
		}
		return true
	default:
		return false
	}
	at := st.highlight
	if at < 0 {
		at = slices.IndexFunc(rows, func(r fontRow) bool { return r.heading == "" && r.value == f.chosen() })
	}
	for at += step; at >= 0 && at < len(rows); at += step {
		if rows[at].heading == "" {
			st.highlight = at
			st.list.ScrollIntoView(at)
			break
		}
	}
	return true
}

func (s *Controller) pickFont(f fontPicker, value string) {
	s.fonts.pick.open = ""
	if *f.choice == value {
		return
	}
	*f.choice = value
	f.onChange()
}

func (s *Controller) fontLine(c *ui.Context, p kit.Palette, f fontPicker, r fontRow, i int, sheet bool) {
	t := c.Theme()
	height := fontRowHeight(r, sheet)
	if r.heading != "" {
		ui.Row(c.Key("heading-"+r.heading)).FillWidth().Height(height).Padding(0, 8, 3, 8).AlignItems(ui.End).Children(func() {
			ui.Text(c, r.heading).FontSize(kit.FontCaption).FontWeight(kit.WeightStrong).TextColor(p.Tertiary).SingleLine()
		})
		return
	}
	on, st, size := r.value == f.chosen(), &s.fonts.pick, kit.FontBody
	row := ui.ButtonBase(c.Key("font-"+r.label)).FillWidth().Height(height).Padding(0, 10, 0, 6).Gap(6).Radius(6).AlignItems(ui.Center).Justify(ui.Start).
		Role(ui.RoleOption).Label(r.label).AccessSelected(on).TabStop(false)
	if sheet {
		size = kit.FontHeading
		row.Radius(10)
	}
	switch {
	case row.Pressed():
		row.Background(p.Pressed)
	case on, st.highlight == i, kit.TouchHover(c, row):
		row.Background(t.Text.Alpha(.08))
	}
	kit.ApplyTouchPressScale(c, row, .985, s.host.MotionDisabled(c))
	row.Children(func() {
		ui.Box(c).Size(14, 14).Shrink(0).Center().Children(func() {
			if on {
				kit.CheckIcon.StandardView(c, t.Accent)
			}
		})
		name := ui.Text(c, r.label).FontSize(size).TextColor(p.Text).SingleLine().Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if font := f.font(r.value); font != "" {
			name.Font(font)
		}
		if f.code {
			// The letters that fonts for code tell apart.
			ui.Text(c, "0O 1lI").Font(f.font(r.value)).FontSize(kit.Smaller(size)).TextColor(p.Tertiary).SingleLine().Shrink(0)
		}
	})
	row.OnClick(func() { s.pickFont(f, r.value) })
}
