package answerview

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"kong/internal/genui/answerui"
	"kong/internal/ui/kit"
)

// drawButton draws a button in the look of Kong's card actions: primary
// filled with the accent, secondary outlined, ghost bare, danger red.
func drawButton(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	label := strings.TrimSpace(n.TextContent())
	if label == "" {
		label = strings.TrimSpace(n.String("label"))
	}
	if label == "" {
		return
	}
	variant := n.String("variant")
	base := float32(30)
	fontSize := v.fs(kit.FontBody)
	if n.String("size") == "sm" || n.String("size") == "small" {
		base, fontSize = 26, v.fs(kit.FontLabel)
	}
	h := v.Host.ControlSize(c, base)
	if v.Scale > 1 {
		h = max(h, base*v.Scale)
	}
	disabled := n.Bool("disabled")
	btn := ui.ButtonBase(c.Key(keys.el("-btn"))).Height(h).Padding(0, 14).Radius(min(h/2, 9)).
		Center().Row().Gap(6).MinWidth(0).Shrink(1).Label(label).Disabled(disabled)
	if v.compact() && variant == "primary" && !v.inRow {
		// The main action of a phone card spans its width.
		btn.FillWidth()
	} else {
		v.inline(btn)
	}
	fg := v.P.Text
	switch variant {
	case "primary", "danger":
		bg := v.P.Accent
		if variant == "danger" {
			bg = toneColor(v.T, v.P, "negative")
		}
		if btn.Pressed() {
			bg = bg.Alpha(0.82)
		}
		btn.Background(bg)
		fg = ui.RGB(255, 255, 255)
	case "ghost":
		fg = v.P.Accent
		switch {
		case btn.Pressed():
			btn.Background(v.P.Accent.Alpha(0.14))
		case kit.TouchHover(c, btn):
			btn.Background(v.P.Accent.Alpha(0.08))
		}
	default:
		btn.Border(0.5, v.Tones.CardBorder)
		switch {
		case btn.Pressed():
			btn.Background(v.P.Text.Alpha(0.09))
		case kit.TouchHover(c, btn):
			btn.Background(v.P.Text.Alpha(0.05))
		default:
			btn.Background(v.P.Text.Alpha(0.02))
		}
	}
	if disabled {
		btn.Opacity(0.45)
	}
	icon, hasIcon := icons[strings.ToLower(n.String("icon"))]
	btn.Children(func() {
		if hasIcon {
			icon.StandardView(c, fg)
		}
		txt := ui.Text(c, label).FontSize(fontSize).FontWeight(kit.WeightMedium).TextColor(fg).SingleLine().Ellipsis("…")
		v.noteCut(c, txt, "The button", label, fontSize, kit.WeightMedium)
	})
	btn.OnClick(func() {
		if dispatch(v, n, "onPress", nil) {
			v.Host.HapticSelection(c)
		}
	})
}

// drawFieldLabel shows a control's label above it.
func drawFieldLabel(c *ui.Context, v View, label string) {
	if label = strings.TrimSpace(label); label != "" {
		ui.Text(c, label).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(v.Tones.Secondary)
	}
}

func drawInput(c *ui.Context, v View, n *answerui.Node, keys blockKeys, multiline bool) {
	ctl := v.State.control(keys.State, func(ctl *control) { ctl.text = n.String("defaultValue") })
	ctl.adopt(n.Props["value"], n.Has("value"), func(p any) { ctl.text = n.String("value") })
	label := n.String("label")
	ui.Column(c.Key(keys.el("-field"))).FillWidth().MinWidth(0).Gap(5).Children(func() {
		drawFieldLabel(c, v, label)
		var in ui.Element
		if multiline {
			rows := float32(3)
			if r, ok := n.Number("rows"); ok && r >= 1 {
				rows = float32(min(r, 20))
			}
			line := v.fs(kit.FontBody) * 1.5
			in = kit.SettingsTextArea(c, keys.el("-input"), &ctl.text, label, rows*line+16, max(rows, 8)*line+16)
		} else {
			in = kit.SettingsTextField(c, keys.el("-input"), &ctl.text, label, n.String("placeholder"), 0).FillWidth()
			switch strings.ToLower(strings.TrimSpace(n.String("type"))) {
			case "password":
				in.Password()
			case "number":
				in.Keyboard(ui.KeyboardDecimal)
			case "email":
				in.Keyboard(ui.KeyboardEmail)
			case "tel":
				in.Keyboard(ui.KeyboardPhone)
			case "url":
				in.Keyboard(ui.KeyboardURL)
			}
		}
		if multiline {
			in.Placeholder(n.String("placeholder"))
		}
		in.OnChange(func() { dispatch(v, n, "onChange", ctl.text) })
		if !multiline {
			in.OnSubmit(func() { dispatch(v, n, "onSubmit", ctl.text) })
		}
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

func drawSelect(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	opts := optionsOf(n)
	if len(opts) == 0 {
		return
	}
	ctl := v.State.control(keys.State, func(ctl *control) { ctl.text = opts[0].value })
	ctl.adopt(n.Props["value"], n.Has("value"), func(any) { ctl.text = n.String("value") })
	choices := make([]kit.SelectOption, len(opts))
	for i, o := range opts {
		choices[i] = kit.SelectOption{Value: o.value, Label: o.label}
	}
	ui.Column(c.Key(keys.el("-field"))).FillWidth().MinWidth(0).Gap(5).AlignItems(ui.Start).Children(func() {
		drawFieldLabel(c, v, n.String("label"))
		before := ctl.text
		kit.SettingsSelect(c.Key(keys.el("-select")), &ctl.text, choices)
		if ctl.text != before {
			dispatch(v, n, "onChange", ctl.text)
		}
	})
}

// drawToggle draws a Toggle as a switch beside its label, a Checkbox as a
// box before it; the whole row is the target.
func drawToggle(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	ctl := v.State.control(keys.State, func(ctl *control) { ctl.on = n.Bool("defaultChecked") })
	ctl.adopt(n.Props["checked"], n.Has("checked"), func(any) { ctl.on = n.Bool("checked") })
	label := strings.TrimSpace(n.String("label"))
	if label == "" {
		label = strings.TrimSpace(n.TextContent())
	}
	isSwitch := n.Type == "Toggle"
	padY := float32(4)
	if v.Touch {
		padY = 8
	}
	btn := ui.ButtonBase(c.Key(keys.el("-toggle"))).FillWidth().MinWidth(0).Padding(padY, 2).Radius(7).
		Row().Gap(10).AlignItems(ui.Center).Label(label).Checked(ctl.on)
	if isSwitch {
		btn.Role(ui.RoleSwitch)
	} else {
		btn.Role(ui.RoleCheckBox)
	}
	if v.Touch {
		btn.MinHeight(kit.MinTouchTarget)
	}
	on := ctl.on
	btn.Children(func() {
		if !isSwitch {
			drawCheckBox(c, v, on)
		}
		if label != "" {
			ui.Text(c, label).FontSize(v.fs(kit.FontBody)).TextColor(v.P.Text).Grow(1).Basis(0).MinWidth(0)
		} else {
			ui.Box(c).Grow(1)
		}
		if isSwitch {
			drawSwitch(c, v, on)
		}
	})
	btn.OnClick(func() {
		ctl.on = !ctl.on
		v.Host.HapticSelection(c)
		dispatch(v, n, "onChange", ctl.on)
		v.Host.Invalidate()
	})
}

func drawCheckBox(c *ui.Context, v View, on bool) {
	box := ui.Box(c).Size(17, 17).Radius(5).Border(1, v.P.Text.Alpha(0.3)).Background(v.P.Text.Alpha(0.03)).Center().Shrink(0)
	if on {
		box.Border(1, v.P.Accent).Background(v.P.Accent)
	}
	box.Children(func() {
		if on {
			kit.CheckIcon.StandardView(c, ui.RGB(255, 255, 255))
		}
	})
}

// drawSwitch draws a switch's look; the row around it takes the click.
func drawSwitch(c *ui.Context, v View, on bool) {
	w, h := float32(36), float32(20)
	if v.Touch {
		w, h = 46, 26
	}
	track := v.P.Text.Alpha(0.15)
	if v.T != nil && v.T.Dark {
		track = v.P.Text.Alpha(0.22)
	}
	if on {
		track = v.P.Accent
	}
	ui.Row(c).Size(w, h).Radius(h / 2).Background(track).Padding(2).Shrink(0).
		Justify(map[bool]ui.Align{true: ui.End, false: ui.Start}[on]).Children(func() {
		ui.Box(c).Size(h-4, h-4).Radius((h - 4) / 2).Background(ui.RGB(255, 255, 255))
	})
}

func drawSlider(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	lo, hi := 0.0, 100.0
	if f, ok := n.Number("min"); ok {
		lo = f
	}
	if f, ok := n.Number("max"); ok {
		hi = f
	}
	if hi <= lo {
		hi = lo + 1
	}
	step := 1.0
	if hi-lo <= 10 {
		step = (hi - lo) / 100
	}
	if f, ok := n.Number("step"); ok && f > 0 {
		step = f
	}
	ctl := v.State.control(keys.State, func(ctl *control) { ctl.num = lo })
	ctl.adopt(n.Props["value"], n.Has("value"), func(any) {
		if f, ok := n.Number("value"); ok {
			ctl.num = f
		}
	})
	ctl.num = max(lo, min(hi, ctl.num))
	label := n.String("label")
	ui.Column(c.Key(keys.el("-field"))).FillWidth().MinWidth(0).Gap(4).Children(func() {
		ui.Row(c).FillWidth().MinWidth(0).Gap(8).Children(func() {
			ui.Text(c, label).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).TextColor(v.Tones.Secondary).Grow(1).Basis(0).MinWidth(0)
			ui.Text(c, formatSliderValue(ctl.num, step)+n.String("unit")).FontSize(v.fs(kit.FontLabel)).FontWeight(kit.WeightMedium).
				FontFeatures("tnum").TextColor(v.P.Text).SingleLine()
		})
		sl := kit.KeepSidewaysDrag(ui.Slider(c.Key(keys.el("-slider")), &ctl.num, lo, hi)).Step(step).FillWidth().Label(label)
		sl.OnChange(func() { dispatch(v, n, "onChange", ctl.num) })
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

// drawTabs draws a Tabs' Tab children as a segmented control above the
// chosen tab's content. Its value is the chosen tab's index or title.
func drawTabs(c *ui.Context, v View, n *answerui.Node, keys blockKeys, depth int) {
	var tabs []*answerui.Node
	var labels []string
	for i := range n.Children {
		if ch := &n.Children[i]; ch.Type == "Tab" {
			tabs = append(tabs, ch)
			lbl := strings.TrimSpace(ch.String("title"))
			if lbl == "" {
				lbl = strings.TrimSpace(ch.String("label"))
			}
			if lbl == "" {
				lbl = fmt.Sprintf("%d", len(tabs))
			}
			labels = append(labels, lbl)
		}
	}
	if len(tabs) == 0 {
		return
	}
	ctl := v.State.control(keys.State, nil)
	ctl.adopt(n.Props["value"], n.Has("value"), func(any) {
		if f, ok := n.Number("value"); ok {
			ctl.idx = int(f)
			return
		}
		for i, l := range labels {
			if l == n.String("value") {
				ctl.idx = i
			}
		}
	})
	ctl.idx = max(0, min(len(tabs)-1, ctl.idx))
	ui.Column(c.Key(keys.el("-tabs"))).FillWidth().MinWidth(0).Gap(12).Children(func() {
		before := ctl.idx
		// Every label shows whole: many or long tabs scroll sideways
		// rather than squeezing their labels.
		kit.SegmentedControlFit(c, kit.SegmentedFitOpts{
			Key: keys.el("-seg"), Anim: v.Host.GlideAnim(), PadX: 12, Avail: v.Width, Edge: v.Surface,
		}, &ctl.idx, labels...)
		if ctl.idx != before {
			dispatch(v, n, "onChange", ctl.idx)
		}
		tab := tabs[ctl.idx]
		ui.Column(c.Key(fmt.Sprintf("%s-tab-%d", keys.Elem, ctl.idx))).FillWidth().MinWidth(0).Gap(14).Children(func() {
			drawChildren(c, v, tab.Children, fmt.Sprintf("%s.t%d", keys.State, ctl.idx), depth+1)
		})
	})
}

func drawSegmented(c *ui.Context, v View, n *answerui.Node, keys blockKeys) {
	opts := optionsOf(n)
	if len(opts) == 0 {
		return
	}
	labels := make([]string, len(opts))
	for i, o := range opts {
		labels[i] = o.label
	}
	ctl := v.State.control(keys.State, nil)
	ctl.adopt(n.Props["value"], n.Has("value"), func(any) {
		for i, o := range opts {
			if o.value == n.String("value") {
				ctl.idx = i
			}
		}
	})
	ctl.idx = max(0, min(len(opts)-1, ctl.idx))
	before := ctl.idx
	kit.SegmentedControlFit(c, kit.SegmentedFitOpts{
		Key: keys.el("-seg"), Anim: v.Host.GlideAnim(), PadX: 12, Avail: v.Width, Edge: v.Surface,
	}, &ctl.idx, labels...)
	if ctl.idx != before {
		dispatch(v, n, "onChange", opts[ctl.idx].value)
	}
}
