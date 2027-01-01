package answerview

import (
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
	"kong/internal/ui/live"
)

var white = s.RGB(255, 255, 255)

// buttonLook is the look of Kong's card actions, and the color of what is on
// them: primary filled with the accent, danger with red, ghost bare, any other
// outlined.
func (v View) buttonLook(variant string) (look s.Attr, fg s.Color) {
	switch variant {
	case "primary", "danger":
		bg := v.P.Accent
		if variant == "danger" {
			bg = v.tone("negative")
		}
		return s.Of(s.Background(bg), s.Pressed(s.Background(bg.Alpha(0.82)))), white
	case "ghost":
		return s.Of(kit.Hovered(s.Background(v.P.Accent.Alpha(0.08))), s.Pressed(s.Background(v.P.Accent.Alpha(0.14)))), v.P.Accent
	}
	return s.Of(s.BorderWidth(0.5), s.BorderColor(v.Tones.CardBorder), s.Background(v.P.Text.Alpha(0.02)),
		kit.Hovered(s.Background(v.P.Text.Alpha(0.05))), s.Pressed(s.Background(v.P.Text.Alpha(0.09)))), v.P.Text
}

// buttonHeight is how tall a button for text of the usual size is, base with a
// pointer.
func (v View) buttonHeight(base float32) float32 {
	return max(kit.WorkspaceControlSize(base), base*v.Scale)
}

// buttonWord is what a button says, on one line.
func (v View) buttonWord(what, label string, size float32, fg s.Color) {
	el := ui.Text(label).Style(s.FontSize(size), s.FontWeight(kit.WeightMedium), s.TextColor(fg), s.SingleLine(true), s.MinWidth(0))
	v.noteCut(el, what, label, size, kit.WeightMedium)
}

func (d part) button() {
	label := strings.TrimSpace(d.n.TextContent())
	if label == "" {
		label = strings.TrimSpace(d.n.String("label"))
	}
	if label == "" {
		return
	}
	base, size := float32(30), d.fs(kit.FontBody)
	if d.n.String("size") == "sm" || d.n.String("size") == "small" {
		base, size = 26, d.fs(kit.FontLabel)
	}
	h, variant := d.buttonHeight(base), d.n.String("variant")
	look, fg := d.buttonLook(variant)
	btn := ui.ButtonBase().Label(label).Disabled(d.n.Bool("disabled")).OnClick(func() {
		if d.dispatch("onPress", nil) {
			kit.PlayTouchHapticSelection()
		}
	})
	btn.Style(s.Height(h), s.Padding(0, 14), s.Radius(min(h/2, 9)), s.Gap(6), s.MinWidth(0), s.Shrink(1), look, s.Disabled(s.Opacity(0.225)))
	if variant == "primary" && !d.inRow {
		// The main action of a phone card spans its width.
		btn.Style(live.Style(func() s.Attr {
			if d.compact() {
				return s.Width(s.Fill)
			}
			return d.place()
		}))
	} else {
		btn.Style(d.place())
	}
	btn.Children(func() {
		if icon, ok := icons[strings.ToLower(d.n.String("icon"))]; ok {
			icon.StandardView(fg)
		}
		d.buttonWord("The button", label, size, fg)
	})
}

// labelLook is the small text naming a control.
func (v View) labelLook() s.Attr {
	return s.Of(s.FontSize(v.fs(kit.FontLabel)), s.FontWeight(kit.WeightMedium), s.TextColor(v.Tones.Secondary))
}

// field draws a control under its label.
func (d part) field(align s.Alignment, control func(label string)) {
	label := strings.TrimSpace(d.n.String("label"))
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(5), s.Align(align)).Children(func() {
		if label != "" {
			ui.Text(label).Style(d.labelLook())
		}
		control(label)
	})
}

func (d part) input() {
	text := valueOf(d.State, d.name, d.n.String("defaultValue"), func() (string, bool) {
		n := d.now()
		return n.String("value"), n.Has("value")
	})
	hint := d.n.String("placeholder")
	changed := func() { d.dispatch("onChange", text.Peek()) }
	d.field(s.Stretch, func(label string) {
		if d.n.Type == "TextArea" {
			rows := float32(3)
			if r, ok := d.n.Number("rows"); ok && r >= 1 {
				rows = float32(min(r, 20))
			}
			line := d.fs(kit.FontBody) * 1.5
			kit.SettingsTextArea(d.key("-input"), text, label, rows*line+16, max(rows, 8)*line+16).Placeholder(hint).OnChange(changed)
			return
		}
		in := kit.Sentences(kit.SettingsTextField(d.key("-input"), text, label, hint, 0)).
			OnSubmit(func() { d.dispatch("onSubmit", text.Peek()) }).OnChange(changed)
		switch strings.ToLower(strings.TrimSpace(d.n.String("type"))) {
		case "password":
			in.Password(true)
		case "number":
			in.Keyboard(ui.KeyboardDecimal)
		case "email":
			in.Keyboard(ui.KeyboardEmail)
		case "tel":
			in.Keyboard(ui.KeyboardPhone)
		case "url":
			in.Keyboard(ui.KeyboardURL)
		}
		in.Style(s.Width(s.Fill))
	})
}

// option is one choice of a Select or a Segmented.
type option struct{ value, label string }

// optionsOf reads a control's choices: its options attribute, as names or
// {value, label}, or its Option children.
func optionsOf(n *answerui.Node) []option {
	var out []option
	if list, ok := n.Props["options"].([]any); ok {
		for _, it := range list {
			if m, ok := it.(map[string]any); ok {
				o := answerui.Node{Props: m}
				val, lbl := o.String("value"), o.String("label")
				if lbl == "" {
					lbl = val
				}
				if val == "" {
					val = lbl
				}
				out = append(out, option{val, lbl})
				continue
			}
			o := answerui.Node{Props: map[string]any{"v": it}}
			out = append(out, option{o.String("v"), o.String("v")})
		}
	}
	for i := range n.Children {
		ch := &n.Children[i]
		if ch.Type != "Option" {
			continue
		}
		lbl := strings.TrimSpace(ch.TextContent())
		val := ch.String("value")
		if val == "" {
			val = lbl
		}
		if lbl == "" {
			lbl = val
		}
		out = append(out, option{val, lbl})
	}
	return out
}

func (d part) choice() {
	opts := optionsOf(d.n)
	if len(opts) == 0 {
		return
	}
	value := valueOf(d.State, d.name, opts[0].value, func() (string, bool) {
		n := d.now()
		return n.String("value"), n.Has("value")
	})
	choices := make([]kit.SelectOption, len(opts))
	for i, o := range opts {
		choices[i] = kit.SelectOption{Value: o.value, Label: o.label}
	}
	d.field(s.Start, func(string) {
		kit.SettingsSelect(live.Via(value.Get, func(v string) {
			value.Set(v)
			d.dispatch("onChange", v)
		}), live.Just(choices))
	})
}

// toggle draws a Toggle as a switch beside its label, a Checkbox as a box
// before it; the whole row is the target.
func (d part) toggle() {
	on := valueOf(d.State, d.name, d.n.Bool("defaultChecked"), func() (bool, bool) {
		n := d.now()
		return n.Bool("checked"), n.Has("checked")
	})
	label := strings.TrimSpace(d.n.String("label"))
	if label == "" {
		label = strings.TrimSpace(d.n.TextContent())
	}
	btn := ui.ButtonBase().Label(label).Checked(on.Get).OnClick(func() {
		on.Set(!on.Peek())
		kit.PlayTouchHapticSelection()
		d.dispatch("onChange", on.Peek())
	})
	btn.Style(s.Width(s.Fill), s.MinWidth(0), s.Padding(4, 2), s.Radius(7), s.Gap(10), s.Justify(s.Start))
	if d.Touch {
		btn.Style(s.PaddingY(8), s.MinHeight(kit.MinTouchTarget))
	}
	words := func() {
		ui.Text(label).Style(s.FontSize(d.fs(kit.FontBody)), s.TextColor(d.P.Text), s.Grow(1), s.Basis(0), s.MinWidth(0))
	}
	if d.n.Type == "Toggle" {
		btn.Role(ui.RoleSwitch).Children(func() {
			words()
			d.switchMark(on.Get)
		})
		return
	}
	btn.Role(ui.RoleCheckBox).Children(func() {
		d.checkMark(on.Get, d.P.Text.Alpha(0.3), d.P.Text.Alpha(0.03), func() { kit.CheckIcon.StandardView(white) })
		words()
	})
}

// checkMark draws a checkbox's look, with mark while it is on; the row around
// it takes the click.
func (v View) checkMark(on func() bool, edge, fill s.Color, mark func()) {
	ui.Box().Style(s.Width(17), s.Height(17), s.Radius(5), s.BorderWidth(1), s.BorderColor(edge), s.Background(fill),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.When(on, s.BorderColor(v.P.Accent), s.Background(v.P.Accent))).Children(func() { ui.Show(on, mark) })
}

// switchMark draws a switch's look; the row around it takes the click.
func (v View) switchMark(on func() bool) {
	w, h := float32(36), float32(20)
	if v.Touch {
		w, h = 46, 26
	}
	track := v.P.Text.Alpha(0.15)
	if v.T.Dark {
		track = v.P.Text.Alpha(0.22)
	}
	ui.Row().Style(s.Width(w), s.Height(h), s.Radius(h/2), s.Background(track), s.Padding(2), s.NoShrink(true),
		s.When(on, s.Background(v.P.Accent), s.Justify(s.End))).Children(func() {
		ui.Box().Style(s.Width(h-4), s.Height(h-4), s.Radius((h-4)/2), s.Background(white))
	})
}

func (d part) slider() {
	lo, hi := 0.0, 100.0
	if f, ok := d.n.Number("min"); ok {
		lo = f
	}
	if f, ok := d.n.Number("max"); ok {
		hi = f
	}
	if hi <= lo {
		hi = lo + 1
	}
	step := 1.0
	if hi-lo <= 10 {
		step = (hi - lo) / 100
	}
	if f, ok := d.n.Number("step"); ok && f > 0 {
		step = f
	}
	value := valueOf(d.State, d.name, lo, func() (float64, bool) { return d.now().Number("value") })
	live.Sync(func() { value.Set(max(lo, min(hi, value.Peek()))) })
	label, unit := d.n.String("label"), d.n.String("unit")
	ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(4)).Children(func() {
		ui.Row().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(8)).Children(func() {
			ui.Text(label).Style(d.labelLook(), s.Grow(1), s.Basis(0), s.MinWidth(0))
			ui.Text(func() string { return formatSliderValue(value.Get(), step) + unit }).
				Style(d.labelLook(), s.FontFeatures("tnum"), s.TextColor(d.P.Text), s.SingleLine(true))
		})
		// 20 high, it has no tick marks.
		ui.StepSlider(value, lo, hi, step).Label(label).OnChange(func() { d.dispatch("onChange", value.Peek()) }).Style(s.Width(s.Fill), s.Height(20))
	})
}

// formatSliderValue shows a slider's value to its step's precision, with
// thousands separated from five digits up so a year such as 2024 stays whole.
func formatSliderValue(f, step float64) string {
	decimals := 0
	if step > 0 && step < 1 {
		_, frac, _ := strings.Cut(strconv.FormatFloat(step, 'f', -1, 64), ".")
		decimals = len(frac)
	}
	num := strconv.FormatFloat(f, 'f', min(decimals, 4), 64)
	if math.Abs(f) >= 10000 {
		num = groupChartDigits(num)
	}
	return num
}

// tabNames are the titles of a Tabs' Tab children.
func (d part) tabNames() (names []string) {
	all := d.children()
	for i := range all {
		if all[i].Type != "Tab" {
			continue
		}
		name := strings.TrimSpace(all[i].String("title"))
		if name == "" {
			name = strings.TrimSpace(all[i].String("label"))
		}
		if name == "" {
			name = strconv.Itoa(len(names) + 1)
		}
		names = append(names, name)
	}
	return names
}

// tabBody is what the i-th Tab child holds.
func (d part) tabBody(i int) []answerui.Node {
	all := d.children()
	for j := range all {
		if all[j].Type == "Tab" {
			if i == 0 {
				return all[j].Children
			}
			i--
		}
	}
	return nil
}

// tabs draws a Tabs' Tab children as a segmented control above the chosen
// tab's content. Its value is the chosen tab's index or title.
func (d part) tabs() {
	live.From(d.tabNames, func(names []string) {
		if len(names) == 0 {
			return
		}
		at := d.pickOf(len(names), func(n *answerui.Node) int {
			if f, ok := n.Number("value"); ok {
				return int(f)
			}
			return slices.Index(names, n.String("value"))
		})
		ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(12)).Children(func() {
			d.segments(at, names, func(i int) any { return i })
			ui.DynamicOn(at.Get, func(i int) {
				ui.Column().Style(s.Width(s.Fill), s.MinWidth(0), s.Gap(14)).Children(func() {
					drawChildren(d.View, func() []answerui.Node { return d.tabBody(i) }, fmt.Sprintf("%s.t%d", d.name, i), d.depth+1)
				})
			})
		})
	})
}

func (d part) segmented() {
	opts := optionsOf(d.n)
	if len(opts) == 0 {
		return
	}
	names := make([]string, len(opts))
	for i, o := range opts {
		names[i] = o.label
	}
	at := d.pickOf(len(opts), func(n *answerui.Node) int {
		value := n.String("value")
		return slices.IndexFunc(opts, func(o option) bool { return o.value == value })
	})
	d.segments(at, names, func(i int) any { return opts[i].value })
}

// pickOf is which one of n the part shows. named finds the one the program's
// value names, -1 for none.
func (d part) pickOf(n int, named func(*answerui.Node) int) *ui.Signal[int] {
	at := valueOf(d.State, d.name, 0, func() (int, bool) {
		now := d.now()
		if !now.Has("value") {
			return 0, false
		}
		i := named(now)
		return min(i, n-1), i >= 0
	})
	live.Sync(func() { at.Set(min(at.Peek(), n-1)) })
	return at
}

// segments draws the segmented control that picks one of names, and tells the
// program the value of the one a person picks. Every name shows whole: many or
// long ones scroll sideways rather than squeezing.
func (d part) segments(at *ui.Signal[int], names []string, value func(int) any) {
	kit.SegmentedControlFit(kit.SegmentedFitOpts{
		Key: d.key("-seg"), Anim: kit.MotionScrollGlideAnimForMode(kit.MotionContextMode()), PadX: 12, Avail: d.Width, Edge: d.Surface,
	}, live.Via(at.Get, func(i int) {
		at.Set(i)
		d.dispatch("onChange", value(i))
	}), names...)
}
